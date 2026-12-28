package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type spendingSession struct {
	t      *testing.T
	db     *gorm.DB
	api    http.Handler
	cookie *http.Cookie
}

func newSpendingSession(t *testing.T, db *gorm.DB, user *model.User) *spendingSession {
	t.Helper()
	const password = "synthetic-spending-test-password"
	hash, err := testutil.PasswordHash(password)
	if err != nil {
		t.Fatal(err)
	}
	user.PasswordHash = hash
	if err := db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	api := router.New(config.Config{SessionSecret: "isolated-spending-test"}, db)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signin", strings.NewReader(fmt.Sprintf(`{"email":%q,"password":%q}`, user.Email, password)))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	api.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("signin: %d %s", res.Code, res.Body)
	}
	return &spendingSession{t: t, db: db, api: api, cookie: res.Result().Cookies()[0]}
}

func (s *spendingSession) get(path string, want int) []byte {
	s.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil)
	req.AddCookie(s.cookie)
	res := httptest.NewRecorder()
	s.api.ServeHTTP(res, req)
	if res.Code != want {
		s.t.Fatalf("GET %s: got %d, want %d: %s", path, res.Code, want, res.Body)
	}
	return res.Body.Bytes()
}

func (s *spendingSession) transactionSpending(query string) struct {
	Data          []model.Transaction `json:"data"`
	Total         int64               `json:"total"`
	SpendTotal    string              `json:"spend_total"`
	SpendCurrency string              `json:"spend_currency"`
	SpendComplete bool                `json:"spend_complete"`
} {
	s.t.Helper()
	var out struct {
		Data          []model.Transaction `json:"data"`
		Total         int64               `json:"total"`
		SpendTotal    string              `json:"spend_total"`
		SpendCurrency string              `json:"spend_currency"`
		SpendComplete bool                `json:"spend_complete"`
	}
	if err := json.Unmarshal(s.get("/transactions?"+query, http.StatusOK), &out); err != nil {
		s.t.Fatal(err)
	}
	return out
}

func seedSpendingFixture(t *testing.T, db *gorm.DB, userID, accountID, assetID, categoryID int64, amount string, on time.Time) *model.Transaction {
	t.Helper()
	desc := "synthetic spending row"
	tx := &model.Transaction{UserID: userID, AccountID: accountID, AssetID: assetID, CategoryID: &categoryID,
		Kind: model.KindFlow, Amount: decimal.RequireFromString(amount), TransactionDate: on, Source: "manual", Description: &desc}
	if err := db.Create(tx).Error; err != nil {
		t.Fatal(err)
	}
	return tx
}

func TestTransactionSpendingDrilldown_MatchesReportsAndKeepsQuantities(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	token := fmt.Sprintf("spend-%d", time.Now().UnixNano())
	usd := testutil.LookupUSDAssetID(t, db)
	assets := repository.NewAssetRepository(db)
	stock, err := assets.EnsureBySymbolKind(ctx, "S"+token, model.AssetKindEquity, "Sample shares")
	if err != nil {
		t.Fatal(err)
	}
	user := model.User{Email: token + "@example.test", LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: usd}
	s := newSpendingSession(t, db, &user)
	account := &model.Account{UserID: user.ID, Name: "Synthetic brokerage", InstitutionSlug: "synthetic", AccountType: "investment", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	cat := &model.Category{UserID: &user.ID, Name: "Equity tax", Slug: token + "-tax"}
	otherCat := &model.Category{UserID: &user.ID, Name: "Other", Slug: token + "-other"}
	if err := db.Create(cat).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(otherCat).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Session{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Position{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Account{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Category{})
		db.Unscoped().Delete(&user)
		db.Unscoped().Where("asset_id = ?", stock.ID).Delete(&model.Position{})
		db.Unscoped().Delete(stock)
	})
	day := func(s string) time.Time {
		v, _ := time.Parse("2006-01-02", s)
		return v
	}
	stockTx := seedSpendingFixture(t, db, user.ID, account.ID, stock.ID, cat.ID, "-10", day("2026-05-10"))
	cashTx := seedSpendingFixture(t, db, user.ID, account.ID, usd, cat.ID, "-20", day("2026-05-10"))
	var priceIDs []int64
	insertPrice := func(assetID, quoteID int64, price string, asOf time.Time) {
		p := &model.Price{AssetID: assetID, QuoteAssetID: quoteID, Price: decimal.RequireFromString(price), AsOf: asOf, Source: "test"}
		if err := db.Create(p).Error; err != nil {
			t.Fatal(err)
		}
		priceIDs = append(priceIDs, p.ID)
	}
	t.Cleanup(func() { db.Unscoped().Where("id IN ?", priceIDs).Delete(&model.Price{}) })
	insertPrice(stock.ID, usd, "50", day("2026-05-10"))

	query := fmt.Sprintf("spending=true&category_id=%d&from=2026-05-01&to=2026-05-31", cat.ID)
	got := s.transactionSpending(query)
	if got.SpendTotal != "520" || got.SpendCurrency != "USD" || !got.SpendComplete {
		t.Fatalf("transactions spend = %s %s complete=%v, want 520 USD complete=true", got.SpendTotal, got.SpendCurrency, got.SpendComplete)
	}
	if len(got.Data) != 2 || got.Total != 2 {
		t.Fatalf("rows = %d total = %d, want 2", len(got.Data), got.Total)
	}
	foundStock := false
	for _, row := range got.Data {
		if row.ID == stockTx.ID {
			foundStock = row.AssetID == stock.ID && row.Amount.Equal(decimal.RequireFromString("-10"))
		}
		if row.ID == cashTx.ID && row.AssetID != usd {
			t.Errorf("cash row asset = %d, want USD", row.AssetID)
		}
	}
	if !foundStock {
		t.Fatalf("stock row lost its quantity or asset: %+v", got.Data)
	}

	var report struct {
		Data struct {
			Spending         string `json:"spending"`
			Currency         string `json:"currency"`
			SpendingComplete bool   `json:"spending_complete"`
		} `json:"data"`
	}
	if err := json.Unmarshal(s.get(fmt.Sprintf("/reports/summary?from=2026-05-01&to=2026-06-01&interval=month&category_id=%d", cat.ID), http.StatusOK), &report); err != nil {
		t.Fatal(err)
	}
	if report.Data.Spending != got.SpendTotal || report.Data.Currency != got.SpendCurrency || report.Data.SpendingComplete != got.SpendComplete {
		t.Fatalf("report = %s %s complete=%v, drill-down = %s %s complete=%v", report.Data.Spending, report.Data.Currency, report.Data.SpendingComplete, got.SpendTotal, got.SpendCurrency, got.SpendComplete)
	}

	// The plain list must not carry spending fields.
	var ordinary map[string]any
	if err := json.Unmarshal(s.get(fmt.Sprintf("/transactions?category_id=%d", cat.ID), http.StatusOK), &ordinary); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"spend_total", "spend_currency", "spend_complete"} {
		if _, ok := ordinary[field]; ok {
			t.Errorf("plain list carries %s", field)
		}
	}

	// Without a historical price, the known cash line counts and completeness is false.
	if err := db.Unscoped().Where("id IN ?", priceIDs).Delete(&model.Price{}).Error; err != nil {
		t.Fatal(err)
	}
	priceIDs = nil
	partial := s.transactionSpending(query)
	if partial.SpendTotal != "20" || partial.SpendCurrency != "USD" || partial.SpendComplete {
		t.Fatalf("missing price spend = %s %s complete=%v, want 20 USD complete=false", partial.SpendTotal, partial.SpendCurrency, partial.SpendComplete)
	}
	insertPrice(stock.ID, usd, "50", day("2026-05-10"))

	// Recategorizing the stock row changes both totals on the next read.
	req := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/v1/transactions/%d", stockTx.ID),
		strings.NewReader(fmt.Sprintf(`{"category_id":%d}`, otherCat.ID)))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(s.cookie)
	res := httptest.NewRecorder()
	s.api.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("recategorize: %d %s", res.Code, res.Body)
	}
	after := s.transactionSpending(query)
	if after.SpendTotal != "20" || !after.SpendComplete {
		t.Fatalf("after recategorize old category spend = %s complete=%v, want 20 complete=true", after.SpendTotal, after.SpendComplete)
	}
	moved := s.transactionSpending(fmt.Sprintf("spending=true&category_id=%d&from=2026-05-01&to=2026-05-31", otherCat.ID))
	if moved.SpendTotal != "500" || !moved.SpendComplete {
		t.Fatalf("moved stock spend = %s complete=%v, want 500 complete=true", moved.SpendTotal, moved.SpendComplete)
	}

	// Changing the date to before the only price makes the stock line incomplete.
	req = httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/v1/transactions/%d", stockTx.ID),
		strings.NewReader(`{"transaction_date":"2026-04-30"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(s.cookie)
	res = httptest.NewRecorder()
	s.api.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("change date: %d %s", res.Code, res.Body)
	}
	apr := s.transactionSpending(fmt.Sprintf("spending=true&category_id=%d&from=2026-04-01&to=2026-04-30", otherCat.ID))
	if apr.SpendTotal != "0" || apr.SpendComplete {
		t.Fatalf("no-price month spend = %s complete=%v, want 0 complete=false", apr.SpendTotal, apr.SpendComplete)
	}

	// Currency only affects spending; an unknown symbol uses the book currency.
	var ordinaryCurrency map[string]any
	if err := json.Unmarshal(s.get(fmt.Sprintf("/transactions?category_id=%d&currency=USD", cat.ID), http.StatusOK), &ordinaryCurrency); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"spend_total", "spend_currency", "spend_complete"} {
		if _, ok := ordinaryCurrency[field]; ok {
			t.Errorf("ordinary list with currency carries %s", field)
		}
	}
	fallback := s.transactionSpending(fmt.Sprintf("spending=true&category_id=%d&from=2026-05-01&to=2026-05-31&currency=ZZZ", cat.ID))
	if fallback.SpendTotal != "20" || fallback.SpendCurrency != "USD" || !fallback.SpendComplete {
		t.Fatalf("unknown currency spend = %s %s complete=%v, want 20 USD complete=true", fallback.SpendTotal, fallback.SpendCurrency, fallback.SpendComplete)
	}
}

func TestTransactionSpendingDrilldown_MatchesBudgetCurrencyAndFallback(t *testing.T) {
	db := openTestDB(t)
	token := fmt.Sprintf("budget-spend-%d", time.Now().UnixNano())
	eur := testutil.LookupAssetID(t, db, "EUR", model.AssetKindFiat)
	usd := testutil.LookupUSDAssetID(t, db)
	user := model.User{Email: token + "@example.test", LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: eur}
	s := newSpendingSession(t, db, &user)
	eurAcc := &model.Account{UserID: user.ID, Name: "Euro cash", InstitutionSlug: "synthetic", AccountType: "checking", PrimaryQuoteAssetID: eur, IsActive: true}
	usdAcc := &model.Account{UserID: user.ID, Name: "Dollar cash", InstitutionSlug: "synthetic", AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := db.Create(eurAcc).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(usdAcc).Error; err != nil {
		t.Fatal(err)
	}
	cat := &model.Category{UserID: &user.ID, Name: "Travel", Slug: token + "-travel"}
	if err := db.Create(cat).Error; err != nil {
		t.Fatal(err)
	}
	budget := &model.Budget{UserID: &user.ID, CategoryID: cat.ID, Period: "monthly", Amount: decimal.RequireFromString("100"), IsActive: true}
	if err := db.Create(budget).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.BudgetAmount{BudgetID: budget.ID, Amount: decimal.RequireFromString("100"), EffectiveFrom: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Unscoped().Where("budget_id = ?", budget.ID).Delete(&model.BudgetAmount{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Session{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Position{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Budget{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Account{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Category{})
		db.Unscoped().Delete(&user)
	})
	day := func(s string) time.Time {
		v, _ := time.Parse("2006-01-02", s)
		return v
	}
	seedSpendingFixture(t, db, user.ID, eurAcc.ID, eur, cat.ID, "-30", day("2026-05-10"))
	seedSpendingFixture(t, db, user.ID, usdAcc.ID, usd, cat.ID, "-20", day("2026-05-10"))

	type budgetSpend struct {
		Currency         string `json:"currency"`
		Spent            string `json:"spent"`
		SpendingComplete bool   `json:"spending_complete"`
	}
	readBudget := func() budgetSpend {
		var out struct {
			Data []budgetSpend `json:"data"`
		}
		if err := json.Unmarshal(s.get("/budgets/spend?on=2026-05-10", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Data) != 1 {
			t.Fatalf("budgets = %+v, want one", out.Data)
		}
		return out.Data[0]
	}
	query := fmt.Sprintf("spending=true&category_id=%d&from=2026-05-01&to=2026-05-31", cat.ID)

	// No USD->EUR rate: the budget falls back to USD, reporting only the USD
	// line and marking itself partial. Its drill-down must match in USD.
	b := readBudget()
	if b.Currency != "USD" || b.Spent != "20" || b.SpendingComplete {
		t.Fatalf("fallback budget = %+v, want USD 20 partial", b)
	}
	fallback := s.transactionSpending(query + "&currency=" + b.Currency)
	if fallback.SpendTotal != b.Spent || fallback.SpendCurrency != b.Currency || fallback.SpendComplete != b.SpendingComplete {
		t.Fatalf("fallback drill-down = %s %s complete=%v, want %+v", fallback.SpendTotal, fallback.SpendCurrency, fallback.SpendComplete, b)
	}

	// With USD->EUR on the day the budget reports in EUR; the drill-down matches.
	p := &model.Price{AssetID: usd, QuoteAssetID: eur, Price: decimal.RequireFromString("1.25"), AsOf: day("2026-05-10"), Source: "test"}
	if err := db.Create(p).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(p) })
	b = readBudget()
	if b.Currency != "EUR" || b.Spent != "55" || !b.SpendingComplete {
		t.Fatalf("converted budget = %+v, want EUR 55 complete", b)
	}
	converted := s.transactionSpending(query + "&currency=" + b.Currency)
	if converted.SpendTotal != b.Spent || converted.SpendCurrency != b.Currency || converted.SpendComplete != b.SpendingComplete {
		t.Fatalf("converted drill-down = %s %s complete=%v, want %+v", converted.SpendTotal, converted.SpendCurrency, converted.SpendComplete, b)
	}
	// An old link without currency uses the book currency, which is EUR here.
	oldLink := s.transactionSpending(query)
	if oldLink.SpendTotal != "55" || oldLink.SpendCurrency != "EUR" || !oldLink.SpendComplete {
		t.Fatalf("old link spend = %s %s complete=%v, want 55 EUR complete=true", oldLink.SpendTotal, oldLink.SpendCurrency, oldLink.SpendComplete)
	}
}
