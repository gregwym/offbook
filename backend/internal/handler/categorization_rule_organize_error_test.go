package handler_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestCategorizationRuleApply_OrganizeUnexpectedErrorLogsAndSanitizes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := testutil.OpenTestDB(t)
	svc := service.NewCategorizationRuleService(
		repository.NewCategorizationRuleRepository(g),
		repository.NewCategoryRepository(g),
	).WithBulkApply(repository.NewTransactionRepository(g), g)
	sqlDB, err := g.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	const uid int64 = 7
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), uid))
		c.Next()
	})
	handler.NewCategorizationRuleHandler(svc).Register(api)

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/apply", strings.NewReader(`{"scope":"organize"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "INTERNAL" || strings.TrimSpace(body.Error) == "" {
		t.Fatalf("body = %s, want INTERNAL with non-empty error field", w.Body.String())
	}
	for _, leak := range []string{"sql:", "SELECT", "INSERT", "UPDATE", "database is closed"} {
		if strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(leak)) {
			t.Fatalf("response leaked %q: %s", leak, w.Body.String())
		}
	}
	logText := logs.String()
	if !strings.Contains(logText, "user=7") || !strings.Contains(logText, "sql: database is closed") {
		t.Fatalf("log = %q, want user id and original error text", logText)
	}
}

func TestCategorizationRuleApply_OrganizeSelectionInvalidReturns422(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := testutil.OpenTestDB(t)
	ctx := t.Context()
	usd := testutil.LookupUSDAssetID(t, g)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	user := &model.User{
		Email: "organize-422-" + suffix + "@example.test", PasswordHash: "x", IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	if err := g.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	account := &model.Account{
		UserID: user.ID, Name: "organize-422-" + suffix, InstitutionSlug: "fixture",
		AccountType: "checking", Currency: "USD", PrimaryQuoteAssetID: usd, IsActive: true,
	}
	if err := g.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	desc := "Corner Shop"
	txn := &model.Transaction{
		UserID: user.ID, AccountID: account.ID, AssetID: usd, Kind: model.KindFlow,
		Amount: decimal.NewFromInt(-10), Description: &desc,
		TransactionDate: time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC), Source: "manual",
	}
	if err := g.Create(txn).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, account.ID)
		g.Unscoped().Delete(&model.User{}, user.ID)
	})
	svc := service.NewCategorizationRuleService(
		repository.NewCategorizationRuleRepository(g),
		repository.NewCategoryRepository(g),
	).WithBulkApply(repository.NewTransactionRepository(g), g)
	preview, err := svc.Organize(ctx, user.ID, true, service.PatternRequest{})
	if err != nil || len(preview.Groups) != 1 {
		t.Fatalf("preview = %+v err=%v", preview, err)
	}
	key := preview.Groups[0].Key
	payload, _ := json.Marshal(map[string]any{
		"scope": "organize", "selected": []string{key}, "choices": map[string]int64{key: -999},
	})
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), user.ID))
		c.Next()
	})
	handler.NewCategorizationRuleHandler(svc).Register(api)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/apply", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "ORGANIZE_SELECTION_INVALID" || !strings.Contains(body.Error, "CORNER SHOP") || !strings.Contains(body.Error, "not available") {
		t.Fatalf("body = %s, want ORGANIZE_SELECTION_INVALID naming group and reason", w.Body.String())
	}
	got := &model.Transaction{}
	if err := g.First(got, txn.ID).Error; err != nil || got.CategoryID != nil {
		t.Fatalf("invalid selection changed row: %+v err=%v", got, err)
	}
}
