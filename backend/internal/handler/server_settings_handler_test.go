package handler_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestServerSettings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := testutil.OpenTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	email := func(name string) string { return fmt.Sprintf("%s-%d@example.test", name, time.Now().UnixNano()) }
	seed := func(name string, admin bool) int64 {
		u := model.User{
			Email: email(name), PasswordHash: "x", IsAdmin: admin,
			PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, g), LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
		}
		if err := g.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	admin, member := seed("admin", true), seed("member", false)
	config, users := repository.NewInstanceConfigRepository(g), repository.NewUserRepository(g)
	if err := config.Upsert(t.Context(), &model.InstanceConfig{SignupMode: model.SignupModeInviteOnly}); err != nil {
		t.Fatal(err)
	}
	user := admin
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), user))
		c.Next()
	})
	handler.NewServerSettingsHandler(service.NewServerSettingsService(config, users)).Register(api)
	expect := func(as int64, method, body string, code int, want string) {
		t.Helper()
		user = as
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1/server/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s %s: status=%d body=%s", method, body, w.Code, w.Body.String())
		}
	}
	signup := func() error {
		svc := auth.NewService(users, repository.NewSessionRepository(g), config, "test-secret-do-not-use-in-prod")
		_, err := svc.Signup(t.Context(), auth.SignupInput{Email: email("new"), Password: "a-strong-password"})
		return err
	}

	expect(admin, http.MethodGet, "", http.StatusOK, `{"can_manage":true,"auto_price_refresh":false,"signup_mode":"invite_only"}`)
	if err := signup(); !errors.Is(err, auth.ErrSignupClosed) {
		t.Fatalf("sign-up by invitation only: %v", err)
	}
	expect(admin, http.MethodPatch, `{"signup_mode":"anyone"}`, http.StatusBadRequest, "INVALID_SIGNUP_MODE")
	expect(admin, http.MethodPatch, `{}`, http.StatusBadRequest, "INVALID_REQUEST")
	expect(admin, http.MethodPatch, `{"auto_price_refresh":true}`, http.StatusOK, `"auto_price_refresh":true,"signup_mode":"invite_only"`)
	expect(admin, http.MethodPatch, `{"signup_mode":"local_multi_tenant"}`, http.StatusOK, `"auto_price_refresh":true,"signup_mode":"local_multi_tenant"`)
	if err := signup(); err != nil {
		t.Fatalf("open sign-up: %v", err)
	}

	expect(member, http.MethodPatch, `{"auto_price_refresh":false}`, http.StatusForbidden, "ADMIN_REQUIRED")
	expect(member, http.MethodGet, "", http.StatusOK, `{"can_manage":false,"auto_price_refresh":true,"signup_mode":"local_multi_tenant"}`)
}
