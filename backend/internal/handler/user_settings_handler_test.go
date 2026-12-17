package handler_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// TestUserSettingsHandlerRejectsLegacyAIWrites covers #960's old-client guard:
// /me/settings only keeps non-AI preferences, and retired per-user AI fields
// return a refresh-required conflict without writing anything.
func TestUserSettingsHandlerRejectsLegacyAIWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), 7))
		c.Next()
	})
	h := handler.NewUserSettingsHandler(service.NewUserSettingsService(nil, nil))
	h.Register(api)

	for _, body := range []string{
		`{"preferred_provider":"openai","api_token":"old"}`,
		`{"preferred_model":"gpt-6-luna"}`,
		`{"auto_categorize":true,"confirm_categorization":true}`,
		`{"reasoning_effort":"high"}`,
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/me/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"SETTINGS_REFRESH_REQUIRED"`) {
			t.Fatalf("PATCH %s: status=%d body=%s", body, w.Code, w.Body.String())
		}
	}

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/me/settings/models", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("old model route status=%d, want 404", w.Code)
	}
}
