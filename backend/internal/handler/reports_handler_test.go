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

// TestReports_InvalidRequestsAreRejected covers the query parsing and
// validation of the three Reports routes before any data is read.
func TestReports_InvalidRequestsAreRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), 7))
		c.Next()
	})
	handler.NewReportsHandler(service.NewDashboardService(nil, nil), handler.NewBooks(noHousehold)).Register(api)

	const span = "from=2026-05-01&to=2026-06-01&interval=month"
	cases := []struct{ name, path, code string }{
		{"summary missing days", "/reports/summary?interval=month", "INVALID_REQUEST"},
		{"summary missing from", "/reports/summary?to=2026-06-01&interval=month", "INVALID_REQUEST"},
		{"summary missing to", "/reports/summary?from=2026-05-01&interval=month", "INVALID_REQUEST"},
		{"summary malformed from", "/reports/summary?from=2026-13-01&to=2026-06-01&interval=month", "INVALID_REQUEST"},
		{"summary malformed to", "/reports/summary?from=2026-05-01&to=nope&interval=month", "INVALID_REQUEST"},
		{"summary ends first", "/reports/summary?from=2026-06-01&to=2026-05-01&interval=month", "INVALID_REQUEST"},
		{"summary missing interval", "/reports/summary?from=2026-05-01&to=2026-06-01", "INVALID_REQUEST"},
		{"summary bad interval", "/reports/summary?from=2026-05-01&to=2026-06-01&interval=hour", "INVALID_REQUEST"},
		{"summary total interval is output only", "/reports/summary?from=2026-05-01&to=2026-06-01&interval=total", "INVALID_REQUEST"},
		{"summary bad group", "/reports/summary?" + span + "&group_by=tag", "INVALID_REQUEST"},
		{"summary bad account id", "/reports/summary?" + span + "&account_id=all", "INVALID_REQUEST"},
		{"summary zero account id", "/reports/summary?" + span + "&account_id=0", "INVALID_REQUEST"},
		{"summary bad category list", "/reports/summary?" + span + "&category_id=1,two", "INVALID_REQUEST"},
		{"summary bad uncategorized", "/reports/summary?" + span + "&uncategorized=maybe", "INVALID_REQUEST"},
		{"summary bad scope", "/reports/summary?" + span + "&scope=everyone", "INVALID_SCOPE"},
		{"options bad scope", "/reports/options?scope=everyone", "INVALID_SCOPE"},
		{"options no household", "/reports/options?scope=household", "NO_HOUSEHOLD"},
		{"transactions bad scope", "/reports/transactions?" + span + "&direction=spending&scope=everyone", "INVALID_SCOPE"},
		{"transactions missing direction", "/reports/transactions?" + span, "INVALID_REQUEST"},
		{"transactions missing from", "/reports/transactions?to=2026-06-01&direction=spending", "INVALID_REQUEST"},
		{"transactions missing to", "/reports/transactions?from=2026-05-01&direction=spending", "INVALID_REQUEST"},
		{"transactions bad direction", "/reports/transactions?" + span + "&direction=all", "INVALID_REQUEST"},
		{"transactions bad group", "/reports/transactions?" + span + "&direction=spending&group_by=tag", "INVALID_REQUEST"},
		{"transactions bad group key", "/reports/transactions?" + span + "&direction=spending&group_key=account:1", "INVALID_REQUEST"},
		{"transactions bad account filter", "/reports/transactions?" + span + "&direction=spending&account_id=x", "INVALID_REQUEST"},
		{"transactions bad uncategorized", "/reports/transactions?" + span + "&direction=spending&uncategorized=yes", "INVALID_REQUEST"},
		{"transactions bad limit", "/reports/transactions?" + span + "&direction=spending&limit=all", "INVALID_REQUEST"},
		{"transactions negative limit", "/reports/transactions?" + span + "&direction=spending&limit=-1", "INVALID_REQUEST"},
		{"transactions bad offset", "/reports/transactions?" + span + "&direction=spending&offset=-2", "INVALID_REQUEST"},
		{"transactions malformed from", "/reports/transactions?from=2026-05-99&to=2026-06-01&direction=spending", "INVALID_REQUEST"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1"+tc.path, nil))
			wantStatus := http.StatusBadRequest
			if tc.code == "NO_HOUSEHOLD" {
				wantStatus = http.StatusForbidden
			}
			if w.Code != wantStatus || codeOf(t, w.Body.Bytes()) != tc.code {
				t.Errorf("GET %s: HTTP %d %s, want %d %s", tc.path, w.Code, w.Body, wantStatus, tc.code)
			}
		})
	}
}
