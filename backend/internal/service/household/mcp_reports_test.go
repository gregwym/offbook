package household_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type mcpBearer string

func (b mcpBearer) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func TestMCPReports_MemberBooks(t *testing.T) {
	households, _, db := newSvc(t)
	owner := seedUser(t, db, "mcp-owner")
	reader := seedUser(t, db, "mcp-reader")
	family := seedHouseholdRow(t, db, owner, "MCP", 30)
	addMember(t, db, family.ID, owner, model.RoleOwner, nil)
	membership := addMember(t, db, family.ID, reader, model.RoleContributor, nil)
	usd := testutil.LookupUSDAssetID(t, db)
	jpy := testutil.LookupAssetID(t, db, "JPY", "fiat")
	shared := seedAccount(t, db, owner, "shared dollars")
	own := seedAccount(t, db, reader, "shared yen")
	balance := seedAccount(t, db, owner, "balance only")
	private := seedAccount(t, db, owner, "private")
	if err := db.Model(own).Update("primary_quote_asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}
	own.PrimaryQuoteAssetID = jpy
	setShare(t, db, shared.ID, family.ID, model.VisibilityBalanceAndTxns)
	setShare(t, db, own.ID, family.ID, model.VisibilityBalanceAndTxns)
	setShare(t, db, balance.ID, family.ID, model.VisibilityBalanceOnly)
	upsertPosition(t, db, shared.UserID, shared.ID, usd, "100")
	upsertPosition(t, db, own.UserID, own.ID, jpy, "1000")
	upsertPosition(t, db, balance.UserID, balance.ID, usd, "50")
	upsertPosition(t, db, private.UserID, private.ID, usd, "9000")
	day := recentInCurrentMonth(time.Now().UTC())
	category := model.Category{Name: "MCP meals", Slug: "mcp-test-meals"}
	if err := db.Create(&category).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&category) })
	monthStart := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC)
	previousMonth := monthStart.AddDate(0, -1, 0)
	for _, b := range []*model.Budget{
		{UserID: &reader, CategoryID: category.ID, Amount: decimal.NewFromInt(100), Period: "monthly", IsActive: true},
		{HouseholdID: &family.ID, CategoryID: category.ID, Amount: decimal.NewFromInt(100), Period: "monthly", IsActive: true},
	} {
		if err := db.Create(b).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(b) })
		for date, amount := range map[time.Time]int64{previousMonth: 80, monthStart: 100} {
			change := &model.BudgetAmount{BudgetID: b.ID, EffectiveFrom: date, Amount: decimal.NewFromInt(amount)}
			if err := db.Create(change).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Delete(change) })
		}
	}
	annualCategory := model.Category{Name: "Annual dues", Slug: "mcp-test-annual-dues"}
	if err := db.Create(&annualCategory).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&annualCategory) })
	for _, b := range []*model.Budget{
		{UserID: &reader, CategoryID: annualCategory.ID, Amount: decimal.NewFromInt(1000), Period: "annual", IsActive: true},
		{HouseholdID: &family.ID, CategoryID: annualCategory.ID, Amount: decimal.NewFromInt(1000), Period: "annual", IsActive: true},
	} {
		if err := db.Create(b).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(b) })
	}
	seedTxn(t, db, owner, shared.ID, "-20", &category.ID, day)
	seedTxn(t, db, owner, private.ID, "-900", &category.ID, day)
	seedTxn(t, db, owner, balance.ID, "-500", &category.ID, day)
	for _, amount := range []string{"-1000", "200"} {
		tx := &model.Transaction{UserID: reader, AccountID: own.ID, CategoryID: &category.ID, AssetID: jpy, Source: "manual", TransactionDate: day, Amount: decimal.RequireFromString(amount)}
		if err := db.Create(tx).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(tx) })
	}
	cfg := config.Config{SessionSecret: "isolated-test-session-secret", FrontendURL: "http://localhost"}
	engine := router.New(cfg, db)
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)
	keyRequest := readKeySession(t, db, engine, cfg.SessionSecret, reader)
	client := func(token string) *mcp.ClientSession {
		t.Helper()
		cc := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		cs, err := cc.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL + "/api/v1/mcp", HTTPClient: &http.Client{Transport: mcpBearer(token)}, MaxRetries: -1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}
	callWith := func(cs *mcp.ClientSession, name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s read failed: %v", name, err)
		}
		row, ok := res.StructuredContent.(map[string]any)
		if !ok {
			t.Fatalf("%s: missing structured content", name)
		}
		return row
	}
	call := func(cs *mcp.ClientSession, name string) map[string]any {
		t.Helper()
		return callWith(cs, name, map[string]any{})
	}
	check := func(name string, row, want map[string]any) {
		t.Helper()
		for key, value := range want {
			if row[key] != value {
				t.Errorf("%s.%s=%v (%T), want %v", name, key, row[key], row[key], value)
			}
		}
		t.Logf("%s: %v", name, want)
	}
	refused := func(cs *mcp.ClientSession) {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "overview", Arguments: map[string]any{}})
		if err == nil || !strings.Contains(err.Error(), http.StatusText(http.StatusUnauthorized)) || res != nil {
			t.Fatalf("old session: expected HTTP 401, got %v", err)
		}
	}
	personal := client(keyRequest(http.MethodPut, "personal", 200))
	insertPrice(t, db, jpy, usd, "0.01", day.UTC().Truncate(24*time.Hour).Add(-time.Hour))
	check("personal overview", call(personal, "overview"), map[string]any{"book": "personal", "spending": "8", "currency": "USD", "net_worth": "10", "flow_complete": true})
	check("personal budgets", call(personal, "budgets"), map[string]any{"book": "personal", "budgeted": "100", "spent_in_budgets": "8", "remaining": "92", "spending_complete": true})
	perHoldings := call(personal, "holdings")
	check("personal holdings", perHoldings, map[string]any{"book": "personal"})
	perHold := perHoldings["holdings"].([]any)
	if len(perHold) != 1 {
		t.Fatalf("personal positions=%v", perHold)
	}
	check("personal holding", perHold[0].(map[string]any), map[string]any{"symbol": "JPY", "quantity": "1000", "value": "10", "complete": true})
	observation := model.AccountBalanceObservation{
		UserID: reader, AccountID: own.ID, AssetID: jpy, Source: "plaid",
		ObservedQuantity: decimal.NewFromInt(1000), AsOf: time.Now().UTC().AddDate(0, 0, -7),
	}
	if err := db.Create(&observation).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Delete(&observation) })
	health := call(personal, "data_health")
	check("personal data health", health, map[string]any{"book": "personal"})
	if len(health["personal_accounts"].([]any)) != 1 {
		t.Fatal("unexpected personal accounts")
	}
	check("personal observation date", health["personal_accounts"].([]any)[0].(map[string]any), map[string]any{"last_observed_on": observation.AsOf.Format(time.DateOnly)})
	generatedAt, _ := health["generated_at"].(string)
	generated, err := time.Parse(time.RFC3339Nano, generatedAt)
	if err != nil || !generated.After(observation.AsOf) {
		t.Fatalf("report generation time %q must follow the stored observation", generatedAt)
	}
	broker, item := pendingPortfolio(t, db, reader)
	check("personal awaiting holdings", call(personal, "overview"), map[string]any{"net_worth": "10", "net_worth_complete": false})
	sharedBook := client(keyRequest(http.MethodPut, "household", 200))
	refused(personal)
	check("shared overview", call(sharedBook, "overview"), map[string]any{"book": "household", "spending": "28", "currency": "USD", "net_worth": "160", "flow_complete": true})
	check("shared budgets", call(sharedBook, "budgets"), map[string]any{"book": "household", "budgeted": "100", "spent_in_budgets": "28", "remaining": "72", "spending_complete": true})
	sharedHoldings := call(sharedBook, "holdings")
	check("shared holdings", sharedHoldings, map[string]any{"book": "household"})
	hhHold := sharedHoldings["holdings"].([]any)
	if len(hhHold) != 1 {
		t.Fatalf("shared holdings=%v", hhHold)
	}
	check("shared allocation", hhHold[0].(map[string]any), map[string]any{"kind": "fiat", "value": "160", "complete": true})
	health = call(sharedBook, "data_health")
	if _, ok := health["personal_accounts"]; ok {
		t.Fatal("household returned personal account details")
	}
	check("shared balance checks", health, map[string]any{"book": "household", "account_count": json.Number("3"), "shared_accounts_without_check_date": json.Number("3")})
	check("private pending", call(sharedBook, "overview"), map[string]any{"net_worth": "160", "net_worth_complete": true})
	setShare(t, db, broker.ID, family.ID, model.VisibilityBalanceOnly)
	check("shared pending", call(sharedBook, "overview"), map[string]any{"net_worth": "160", "net_worth_complete": false})
	check("shared pending health", call(sharedBook, "data_health"), map[string]any{"partial_balances": json.Number("1")})
	if err := db.Model(item).Update("last_sync_status", "ok").Error; err != nil {
		t.Fatal(err)
	}
	check("other product synced", call(sharedBook, "overview"), map[string]any{"net_worth": "160", "net_worth_complete": false})
	upsertPosition(t, db, reader, broker.ID, usd, "0")
	check("confirmed zero", call(sharedBook, "overview"), map[string]any{"net_worth": "160", "net_worth_complete": true})
	check("shared zero health", call(sharedBook, "data_health"), map[string]any{"partial_balances": json.Number("0")})
	if err := db.Model(item).Update("last_sync_status", "error").Error; err != nil {
		t.Fatal(err)
	}
	check("failed retry after zero", call(sharedBook, "overview"), map[string]any{"net_worth": "160", "net_worth_complete": true})
	check("failed retry health", call(sharedBook, "data_health"), map[string]any{"partial_balances": json.Number("0")})
	// Balance-only sharing permits totals and their completeness, without asset names.
	unpricedShared := seedAsset(t, db, "MCPBALANCEONLY", model.AssetKindEquity, usd)
	upsertPosition(t, db, owner, balance.ID, unpricedShared, "3")
	partial := call(sharedBook, "overview")
	check("shared partial estimate", partial, map[string]any{"book": "household", "net_worth": "160", "net_worth_complete": false})
	if _, present := partial["missing_prices"]; present {
		t.Fatal("household overview included individual asset details")
	}
	check("previous household budget", callWith(sharedBook, "budgets", map[string]any{"month": previousMonth.Format("2006-01")}), map[string]any{"budgeted": "80", "remaining": "80", "month": previousMonth.Format("2006-01")})
	if err := db.Model(&model.User{}).Where("id = ?", owner).Update("primary_currency_asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}
	insertPrice(t, db, usd, jpy, "100", day.UTC().Truncate(24*time.Hour).Add(-time.Hour))
	check("shared budget after currency switch", call(sharedBook, "budgets"), map[string]any{"currency": "JPY", "budgeted": "10000", "spent_in_budgets": "2800", "remaining": "7200"})
	if err := db.Where("account_id = ? AND household_id = ?", shared.ID, family.ID).Delete(&model.AccountShare{}).Error; err != nil {
		t.Fatal(err)
	}
	check("same key after unsharing", call(sharedBook, "overview"), map[string]any{"currency": "JPY", "spending": "800", "net_worth": "6000"})
	if err := db.Model(membership).Update("left_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	refused(sharedBook)
	keyRequest(http.MethodPut, "household", 403)
	newPersonal := client(keyRequest(http.MethodPut, "personal", 200))
	missing := seedAsset(t, db, "MCPNOPRICE", model.AssetKindEquity, usd)
	upsertPosition(t, db, reader, own.ID, missing, "3")
	view := call(newPersonal, "overview")
	check("partial overview", view, map[string]any{"net_worth": "10", "net_worth_complete": false})
	if prices := view["missing_prices"].([]any); len(prices) != 1 || prices[0] != "MCPNOPRICE" {
		t.Fatal("expected the personal book to name its own unpriced asset")
	}
	rows := call(newPersonal, "holdings")["holdings"].([]any)
	unpriced := 0
	for _, entry := range rows {
		row := entry.(map[string]any)
		if row["complete"] == false && row["value"] == nil && row["quantity"] == "3" {
			unpriced++
		}
	}
	if unpriced != 1 {
		t.Fatal("expected an unpriced position with its quantity and no market value")
	}
	ownerSettings := readKeySession(t, db, engine, cfg.SessionSecret, owner)
	ownerBook := client(ownerSettings(http.MethodPut, "household", http.StatusOK))
	check("owner before dissolution", call(ownerBook, "overview"), map[string]any{"book": "household"})
	if err := households.Dissolve(t.Context(), owner, family.ID); err != nil {
		t.Fatal(err)
	}
	refused(ownerBook)
	check("personal after dissolution", call(newPersonal, "overview"), map[string]any{"book": "personal", "spending": "8"})

	keyRequest(http.MethodDelete, "", 204)
	refused(newPersonal)
}
