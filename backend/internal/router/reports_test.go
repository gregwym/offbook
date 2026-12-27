package router_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/router"
)

// TestReportsRoutes_RequireSession checks that the new Reports routes sit
// behind the existing session middleware like every other report: without a
// signed-in user they answer 401 and read nothing.
func TestReportsRoutes_RequireSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := router.New(config.Config{SessionSecret: "00000000000000000000000000000000", FrontendURL: "http://localhost:5173"}, openTestDB(t))
	for _, path := range []string{
		"/api/v1/reports/summary?from=2026-12-01&to=2027-01-01&interval=month",
		"/api/v1/reports/summary?from=2026-12-01&to=2027-01-01&interval=month&scope=household",
		"/api/v1/reports/options",
		"/api/v1/reports/options?scope=household",
		"/api/v1/reports/transactions?from=2026-12-01&to=2027-01-01&direction=spending",
		"/api/v1/reports/transactions?from=2026-12-01&to=2027-01-01&direction=spending&scope=household",
	} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without session: HTTP %d %s, want 401", path, w.Code, w.Body)
		}
	}
}
