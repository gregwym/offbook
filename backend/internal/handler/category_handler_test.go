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

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// #1164: PATCH /categories/:id stays a partial update and accepts optional
// icon and color. Reads fill a default color; invalid appearance is refused.
func TestCategoryHandler_AppearancePatchContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := testutil.OpenTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	stamp := time.Now().UnixNano()
	usd := testutil.LookupUSDAssetID(t, g)
	mkUser := func(label string, admin bool) int64 {
		u := model.User{Email: fmt.Sprintf("category-handler-%s-%d@example.test", label, stamp), PasswordHash: "x", IsAdmin: admin,
			PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
		if err := g.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	admin, member := mkUser("admin", true), mkUser("member", false)

	var actor int64
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), actor))
		c.Next()
	})
	handler.NewCategoryHandler(service.NewCategoryService(g)).Register(api)

	do := func(method, path, body string, as int64) (int, []byte) {
		t.Helper()
		actor = as
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.Bytes()
	}
	decode := func(body []byte) model.Category {
		t.Helper()
		var env struct {
			Data model.Category `json:"data"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
		return env.Data
	}

	status, body := do(http.MethodPost, "/categories", fmt.Sprintf(`{"name":"Handler Look %d"}`, stamp), admin)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	created := decode(body)
	if created.Color == nil || *created.Color != model.DefaultCategoryColor(created.ID) {
		t.Fatalf("created color = %v, want default %s", created.Color, model.DefaultCategoryColor(created.ID))
	}
	path := fmt.Sprintf("/categories/%d", created.ID)

	status, body = do(http.MethodPatch, path, `{"icon":"plane","color":"#a1b2c3"}`, admin)
	if status != http.StatusOK {
		t.Fatalf("patch appearance = %d %s", status, body)
	}
	got := decode(body)
	if got.Icon == nil || *got.Icon != "plane" || got.Color == nil || *got.Color != "#A1B2C3" {
		t.Fatalf("patched = icon %v color %v", got.Icon, got.Color)
	}

	status, body = do(http.MethodPatch, path, fmt.Sprintf(`{"name":"Handler Renamed %d"}`, stamp), admin)
	if status != http.StatusOK {
		t.Fatalf("name-only patch = %d %s", status, body)
	}
	got = decode(body)
	if got.Icon == nil || *got.Icon != "plane" || got.Color == nil || *got.Color != "#A1B2C3" {
		t.Fatalf("name-only patch changed appearance: icon %v color %v", got.Icon, got.Color)
	}

	for _, tc := range []struct{ body, code string }{
		{`{}`, "INVALID_REQUEST"},
		{`{"icon":"<svg>"}`, "INVALID_ICON"},
		{`{"icon":3}`, "INVALID_ICON"},
		{`{"color":"red"}`, "INVALID_COLOR"},
		{`{"color":"#fff"}`, "INVALID_COLOR"},
		{`{"color":3}`, "INVALID_COLOR"},
	} {
		status, body = do(http.MethodPatch, path, tc.body, admin)
		if status != http.StatusBadRequest || codeOf(t, body) != tc.code {
			t.Errorf("patch %s = %d %s, want 400 %s", tc.body, status, body, tc.code)
		}
	}

	status, body = do(http.MethodPatch, path, `{"icon":null}`, admin)
	if status != http.StatusOK || decode(body).Icon != nil || *decode(body).Color != "#A1B2C3" {
		t.Errorf("clear icon = %d %s", status, body)
	}
	status, body = do(http.MethodPatch, path, `{"color":null}`, admin)
	got = decode(body)
	if status != http.StatusOK || got.Color == nil || *got.Color != model.DefaultCategoryColor(created.ID) {
		t.Errorf("clear color = %d %s, want default", status, body)
	}
	status, body = do(http.MethodPatch, path, `{"icon":"car","color":"#112233"}`, admin)
	if status != http.StatusOK {
		t.Fatalf("re-set = %d %s", status, body)
	}
	status, body = do(http.MethodPatch, path, `{"icon":"","color":""}`, admin)
	got = decode(body)
	if status != http.StatusOK || got.Icon != nil || *got.Color != model.DefaultCategoryColor(created.ID) {
		t.Errorf("clear with empty strings = %d %s", status, body)
	}

	status, body = do(http.MethodPatch, path, `{"color":"#445566"}`, member)
	if status != http.StatusForbidden || codeOf(t, body) != "CATEGORY_ADMIN_REQUIRED" {
		t.Errorf("member patch = %d %s, want 403 CATEGORY_ADMIN_REQUIRED", status, body)
	}
	status, body = do(http.MethodPatch, "/categories/999999999", `{"icon":"car"}`, admin)
	if status != http.StatusNotFound || codeOf(t, body) != "CATEGORY_NOT_FOUND" {
		t.Errorf("unknown patch = %d %s, want 404 CATEGORY_NOT_FOUND", status, body)
	}

	// GET fills a legacy uncolored row's display color for any member.
	legacy := &model.Category{Name: fmt.Sprintf("Handler Legacy %d", stamp), Slug: fmt.Sprintf("handler-legacy-%d", stamp)}
	if err := g.Create(legacy).Error; err != nil {
		t.Fatal(err)
	}
	status, body = do(http.MethodGet, "/categories", "", member)
	if status != http.StatusOK {
		t.Fatalf("list = %d %s", status, body)
	}
	var listed struct {
		Data []model.Category `json:"data"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range listed.Data {
		if c.ID == legacy.ID {
			found = true
			if c.Color == nil || *c.Color != model.DefaultCategoryColor(legacy.ID) {
				t.Errorf("listed legacy color = %v, want default %s", c.Color, model.DefaultCategoryColor(legacy.ID))
			}
		}
	}
	if !found {
		t.Error("legacy category missing from GET /categories")
	}
}
