package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

type stubModelLister struct {
	ids    []string
	err    error
	userID int64
}

func (s *stubModelLister) Models(_ context.Context, userID int64) ([]string, error) {
	s.userID = userID
	return s.ids, s.err
}

// TestUserSettingsModels_Route covers the backend-only model discovery
// endpoint and its single fallback error code (#954).
func TestUserSettingsModels_Route(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name       string
		lister     *stubModelLister
		attach     bool
		wantStatus int
		wantBody   string
	}{
		{"lists saved provider models", &stubModelLister{ids: []string{"gpt-5.6-sol", "gpt-6-luna"}}, true, http.StatusOK, `{"data":{"models":["gpt-5.6-sol","gpt-6-luna"]}}`},
		{"unavailable", &stubModelLister{err: service.ErrModelList}, true, http.StatusBadGateway, `"code":"MODELS_UNAVAILABLE"`},
		{"no lister", nil, false, http.StatusBadGateway, `"code":"MODELS_UNAVAILABLE"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			api := r.Group("/api/v1")
			api.Use(func(c *gin.Context) {
				c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), 7))
				c.Next()
			})
			h := handler.NewUserSettingsHandler(service.NewUserSettingsService(nil, nil))
			if tc.attach {
				h = h.WithModels(tc.lister)
			}
			h.Register(api)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/me/settings/models", nil))
			if w.Code != tc.wantStatus || !strings.Contains(w.Body.String(), tc.wantBody) {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if tc.attach && tc.lister.userID != 7 {
				t.Fatalf("lister user = %d, want session user 7", tc.lister.userID)
			}
		})
	}
}
