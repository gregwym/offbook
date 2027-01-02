package household_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestMain(m *testing.M) { os.Exit(testutil.RunWithTestDB(m)) }

// app is the household service with the reports and plans it feeds, and the
// routes that serve them.
type app struct {
	db         *gorm.DB
	households *household.Service
	reports    *service.DashboardService
	budgets    *service.BudgetService
	goals      *service.SavingsGoalService
	router     *gin.Engine
	api        *gin.RouterGroup
}

func newApp(t *testing.T) *app {
	t.Helper()
	db := testutil.OpenTestDB(t)
	accounts := repository.NewAccountRepository(db)
	values := valuation.NewService(repository.NewPositionRepository(db), repository.NewPriceRepository(db),
		repository.NewAssetRepository(db), accounts)
	a := &app{
		db:         db,
		households: household.NewService(db, "household-test-secret"),
		reports:    service.NewDashboardService(repository.NewDashboardRepository(db), values),
		budgets:    service.NewBudgetService(repository.NewBudgetRepository(db), repository.NewCategoryRepository(db)),
		goals:      service.NewSavingsGoalService(repository.NewSavingsGoalRepository(db), accounts),
		router:     gin.New(),
	}
	a.api = a.router.Group("/api/v1")
	books := handler.NewBooks(a.households.Book)
	handler.NewDashboardHandler(a.reports, books).Register(a.api)
	handler.NewReportsHandler(a.reports, books).Register(a.api)
	handler.NewBudgetHandler(a.budgets, books).Register(a.api)
	handler.NewSavingsGoalHandler(a.goals, books).Register(a.api)
	handler.NewHouseholdHandler(a.households).Register(a.api)
	txSvc := service.NewTransactionService(repository.NewTransactionRepository(db), accounts, repository.NewCategoryRepository(db)).
		WithStatementPositions(db, repository.NewAssetRepository(db))
	handler.NewTransactionHandler(txSvc).WithBooks(books).Register(a.api)
	return a
}

// send makes a request as one user.
func (a *app) send(t *testing.T, userID int64, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	a.router.ServeHTTP(res, req.WithContext(auth.WithUser(t.Context(), userID)))
	return res
}

// get reads a report into out and returns the raw response.
func (a *app) get(t *testing.T, userID int64, path string, out any) string {
	t.Helper()
	res := a.send(t, userID, http.MethodGet, path, "")
	if err := json.Unmarshal(res.Body.Bytes(), &struct{ Data any }{out}); err != nil || res.Code != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d %s", path, res.Code, res.Body)
	}
	return res.Body.String()
}

// family makes a household owned by the first user, with the others in it.
func (a *app) family(t *testing.T, owner int64, contributors ...int64) *model.Household {
	t.Helper()
	h, err := a.households.Create(t.Context(), owner, "Family")
	if err != nil {
		t.Fatal(err)
	}
	for _, userID := range contributors {
		a.join(t, owner, userID, model.RoleContributor)
	}
	return h
}

func (a *app) join(t *testing.T, owner, userID int64, role string) {
	t.Helper()
	invite, err := a.households.CreateInvite(t.Context(), owner, role)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.households.AcceptInvite(t.Context(), userID, invite.Token); err != nil {
		t.Fatal(err)
	}
}

func (a *app) share(t *testing.T, acct *model.Account, visibility string) {
	t.Helper()
	home, err := a.households.Get(t.Context(), acct.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.households.SetShare(t.Context(), acct.UserID, acct.ID, home.Household.ID, visibility); err != nil {
		t.Fatal(err)
	}
}

func create(t *testing.T, db *gorm.DB, row any) {
	t.Helper()
	if err := db.Create(row).Error; err != nil {
		t.Fatal(err)
	}
}

func seedUser(t *testing.T, db *gorm.DB, label string) int64 {
	t.Helper()
	u := &model.User{
		Email:        fmt.Sprintf("hh-%s-%d@example.test", label, time.Now().UnixNano()),
		PasswordHash: "x", LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
		PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, db),
	}
	create(t, db, u)
	return u.ID
}

func setCurrency(t *testing.T, db *gorm.DB, userID, assetID int64) {
	t.Helper()
	if err := db.Model(&model.User{}).Where("id = ?", userID).Update("primary_currency_asset_id", assetID).Error; err != nil {
		t.Fatal(err)
	}
}

func seedAccount(t *testing.T, db *gorm.DB, userID int64, name string) *model.Account {
	t.Helper()
	acct := &model.Account{
		UserID: userID, Name: name, InstitutionSlug: "fixture", AccountType: "checking",
		PrimaryQuoteAssetID: testutil.LookupUSDAssetID(t, db), IsActive: true,
	}
	create(t, db, acct)
	return acct
}

func seedCategory(t *testing.T, db *gorm.DB, name string) *model.Category {
	t.Helper()
	c := &model.Category{Name: name, Slug: fmt.Sprintf("hh-%d", time.Now().UnixNano())}
	create(t, db, c)
	t.Cleanup(func() { db.Unscoped().Delete(c) })
	return c
}

func seedAsset(t *testing.T, db *gorm.DB, symbol, kind string, quoteAssetID int64) int64 {
	t.Helper()
	asset := &model.Asset{Symbol: symbol, Kind: kind, QuoteCurrencyAssetID: &quoteAssetID, Precision: 8}
	create(t, db, asset)
	t.Cleanup(func() { db.Unscoped().Delete(asset) })
	return asset.ID
}

func hold(t *testing.T, db *gorm.DB, acct *model.Account, assetID int64, quantity string) {
	t.Helper()
	err := db.Exec(`
		INSERT INTO positions (user_id, account_id, asset_id, quantity, updated_at)
		VALUES (?, ?, ?, ?, NOW())
		ON CONFLICT (account_id, asset_id) WHERE deleted_at IS NULL
		DO UPDATE SET quantity = EXCLUDED.quantity, updated_at = NOW()
	`, acct.UserID, acct.ID, assetID, decimal.RequireFromString(quantity)).Error
	if err != nil {
		t.Fatal(err)
	}
}

func insertPrice(t *testing.T, db *gorm.DB, assetID, quoteAssetID int64, price string, asOf time.Time) {
	t.Helper()
	row := &model.Price{AssetID: assetID, QuoteAssetID: quoteAssetID, Price: decimal.RequireFromString(price), AsOf: asOf, Source: "test"}
	create(t, db, row)
	t.Cleanup(func() { db.Unscoped().Delete(row) })
}
