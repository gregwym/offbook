package handler_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

// TestCategorizationRuleReorder_RequestValidation covers the branches of
// POST /categorization-rules/reorder (#540) that return before the service
// touches the DB. Order mismatches and tenant isolation are covered by the
// service DB tests.
func TestCategorizationRuleReorder_RequestValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), 7))
		c.Next()
	})
	handler.NewCategorizationRuleHandler(service.NewCategorizationRuleService(nil, nil)).Register(api)

	tests := []struct {
		name, body string
	}{
		{"missing rule_ids", `{}`},
		{"malformed ids", `{"rule_ids":["x"]}`},
		{"not json", `rule_ids=1`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/reorder", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (%s)", w.Code, w.Body.String())
			}
			if got := codeOf(t, w.Body.Bytes()); got != "INVALID_REQUEST" {
				t.Errorf("code = %q, want INVALID_REQUEST", got)
			}
		})
	}
}

// TestCategorizationRuleHandler_IncludeManualContract (#1198): POST /apply
// defaults include_manual to false for old clients and counts only matched
// manual rows; include_manual true previews and applies them. POST /preview
// defaults include_manual to true and an explicit false counts only the
// manual rows the draft wins.
func TestCategorizationRuleHandler_IncludeManualContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testutil.OpenTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	stamp := time.Now().UnixNano()
	usd := testutil.LookupUSDAssetID(t, db)
	user := &model.User{
		Email: fmt.Sprintf("rule-handler-%d@example.test", stamp), PasswordHash: "x",
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	cat := &model.Category{Name: "RuleHandlerChildcare", Slug: fmt.Sprintf("rule-handler-childcare-%d", stamp)}
	if err := db.Create(cat).Error; err != nil {
		t.Fatal(err)
	}
	account := &model.Account{UserID: user.ID, Name: "Rule Handler Checking", InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD"}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	rename := "Birch Tree Academy"
	rule := &model.CategorizationRule{
		UserID: user.ID, Pattern: "Childcare", MatchType: "contains", CategoryID: &cat.ID,
		RenameMerchant: &rename, Priority: 50, IsActive: true,
	}
	if err := db.Create(rule).Error; err != nil {
		t.Fatal(err)
	}
	seed := func(description string) {
		method := "manual"
		row := &model.Transaction{
			UserID: user.ID, AccountID: account.ID, Amount: decimal.NewFromInt(-10),
			TransactionDate: time.Now().UTC(), Source: "manual", Description: &description,
			CategoryID: &cat.ID, CategorizationMethod: &method,
		}
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed transaction: %v", err)
		}
	}
	seed("Childcare Center 1")
	seed("Childcare Center 2")
	seed("Unrelated shop 1")
	seed("Unrelated shop 2")

	svc := service.NewCategorizationRuleService(
		repository.NewCategorizationRuleRepository(db), repository.NewCategoryRepository(db),
	).WithBulkApply(repository.NewTransactionRepository(db), db).WithAccounts(repository.NewAccountRepository(db))
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) { c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), user.ID)) })
	handler.NewCategorizationRuleHandler(svc).Register(api)

	post := func(path, body string) []byte {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST %s = %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	apply := func(body string) service.ApplyResult {
		t.Helper()
		var env struct {
			Data service.ApplyResult `json:"data"`
		}
		if err := json.Unmarshal(post("/categorization-rules/apply", body), &env); err != nil {
			t.Fatalf("decode apply: %v", err)
		}
		return env.Data
	}
	previewDraft := func(body string) service.DraftPreview {
		t.Helper()
		var env struct {
			Data service.DraftPreview `json:"data"`
		}
		if err := json.Unmarshal(post("/categorization-rules/preview", body), &env); err != nil {
			t.Fatalf("decode preview: %v", err)
		}
		return env.Data
	}

	if got := apply(`{}`); got.Updated != 0 || got.SkippedManual != 2 {
		t.Errorf("legacy apply = %+v, want updated 0, skipped_manual 2 (only matched manual rows)", got)
	}
	if got := apply(`{"dry_run":true,"include_manual":true}`); !got.DryRun || got.Updated != 2 || got.Renamed != 2 || got.Recategorized != 0 || got.SkippedManual != 0 {
		t.Errorf("include-manual preview = %+v, want dry_run, updated 2, renamed 2, recategorized 0, skipped_manual 0", got)
	}

	draft := fmt.Sprintf(`{"rule_id":%d,"pattern":"Childcare","match_type":"contains","category_id":%d,"rename_merchant":%q,"priority":50,"is_active":true}`, rule.ID, cat.ID, rename)
	if got := previewDraft(draft); got.Matched != 2 || got.WouldChange != 2 || got.WouldRename != 2 || got.SkippedManual != 0 {
		t.Errorf("default draft preview = %+v, want matched 2, would_change 2, would_rename 2, skipped_manual 0", got)
	}
	excluded := fmt.Sprintf(`{"rule_id":%d,"pattern":"Childcare","match_type":"contains","category_id":%d,"rename_merchant":%q,"priority":50,"is_active":true,"include_manual":false}`, rule.ID, cat.ID, rename)
	if got := previewDraft(excluded); got.Matched != 0 || got.WouldChange != 0 || got.SkippedManual != 2 {
		t.Errorf("excluded draft preview = %+v, want matched 0, would_change 0, skipped_manual 2 (not 4)", got)
	}

	if got := apply(`{"include_manual":true}`); got.Updated != 2 || got.Renamed != 2 || got.SkippedManual != 0 || got.ReceiptID == 0 {
		t.Errorf("include-manual apply = %+v, want updated 2, renamed 2, skipped_manual 0, receipt", got)
	}
	if got := apply(`{"include_manual":true}`); got.Updated != 0 || got.SkippedManual != 0 {
		t.Errorf("re-apply = %+v, want updated 0, skipped_manual 0", got)
	}
}
