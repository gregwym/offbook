package handler_test

import (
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

func TestUserSettingsPriceRefresh(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := testutil.OpenTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	user := model.User{
		Email: "preferences-" + time.Now().Format("150405.000000000") + "@example.test", PasswordHash: "x",
		PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, g), LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	if err := g.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), user.ID))
		c.Next()
	})
	handler.NewUserSettingsHandler(service.NewUserSettingsService(repository.NewUserSettingsRepository(g))).Register(api)
	expect := func(method, body string, code int, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1/me/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s %s: status=%d body=%s", method, body, w.Code, w.Body.String())
		}
	}
	expect(http.MethodGet, "", http.StatusOK, `"auto_price_refresh":false`)
	expect(http.MethodPatch, `{"preferred_model":"old"}`, http.StatusBadRequest, "INVALID_REQUEST")
	expect(http.MethodPatch, `{"auto_price_refresh":true}`, http.StatusOK, `"auto_price_refresh":true`)
	expect(http.MethodGet, "", http.StatusOK, `"auto_price_refresh":true`)
	expect(http.MethodPatch, `{"classification_preferences":" Costco is Groceries. "}`, http.StatusOK, `"auto_price_refresh":true,"classification_preferences":"Costco is Groceries."`)
	expect(http.MethodPatch, `{"auto_price_refresh":false}`, http.StatusOK, `"auto_price_refresh":false`)
	expect(http.MethodGet, "", http.StatusOK, `"auto_price_refresh":false,"classification_preferences":"Costco is Groceries."`)
}
