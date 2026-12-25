package handler_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// TestDashboard_SpanValidation: a report over time says which days or interval
// it cannot use, before it reads anything.
func TestDashboard_SpanValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), 7))
		c.Next()
	})
	handler.NewDashboardHandler(service.NewDashboardService(nil, nil), handler.NewBooks(noHousehold)).Register(api)

	for name, query := range map[string]string{
		"no days":          "interval=day",
		"malformed day":    "from=2026-13-01&to=2026-12-31&interval=day",
		"ends first":       "from=2026-05-02&to=2026-05-01&interval=day",
		"no interval":      "from=2026-05-01&to=2026-05-02",
		"unknown interval": "from=2026-05-01&to=2026-05-02&interval=hour",
		"too many steps":   "from=2016-05-01&to=2026-05-01&interval=day",
	} {
		for _, route := range []string{"cash-flow", "net-worth"} {
			t.Run(route+"/"+name, func(t *testing.T) {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/dashboard/"+route+"?"+query, nil))
				if w.Code != http.StatusBadRequest || codeOf(t, w.Body.Bytes()) != "INVALID_REQUEST" {
					t.Fatalf("HTTP %d %s, want 400 INVALID_REQUEST", w.Code, w.Body)
				}
			})
		}
	}
	for name, query := range map[string]string{
		"malformed day":     "from=2026-13-01",
		"ends first":        "from=2026-05-02&to=2026-05-01",
		"malformed account": "account_id=all",
		"malformed page":    "limit=all",
	} {
		for _, route := range []string{"portfolio", "portfolio/activity"} {
			if name == "malformed page" && route == "portfolio" {
				continue
			}
			t.Run(route+"/"+name, func(t *testing.T) {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/dashboard/"+route+"?"+query, nil))
				if w.Code != http.StatusBadRequest || codeOf(t, w.Body.Bytes()) != "INVALID_REQUEST" {
					t.Fatalf("HTTP %d %s, want 400 INVALID_REQUEST", w.Code, w.Body)
				}
			})
		}
	}
}
