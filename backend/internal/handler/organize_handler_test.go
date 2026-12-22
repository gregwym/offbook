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
	"github.com/gregwym/offbook/backend/internal/service/organize"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestOrganizeHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testutil.OpenTestDB(t)
	off := func(context.Context) (*service.ResolvedProvider, error) { return nil, nil }
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) { c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), 7)) })
	handler.NewOrganizeHandler(organize.New(db, off, nil, organize.Config{})).Register(api)
	for _, tc := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{http.MethodPost, "/organize/apply", "{", http.StatusBadRequest, "INVALID_REQUEST"},
		{http.MethodPost, "/organize/run", `{"everything":true}`, http.StatusConflict, "ANALYSIS_SETTINGS"},
		{http.MethodGet, "/organize/run", "", http.StatusOK, ""},
		{http.MethodDelete, "/organize/run", "", http.StatusOK, ""},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/v1"+tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.status || tc.code != "" && codeOf(t, w.Body.Bytes()) != tc.code {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}
