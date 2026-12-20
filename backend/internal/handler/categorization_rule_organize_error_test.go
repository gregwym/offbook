package handler_test

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestCategorizationRuleApply_OrganizeUnexpectedErrorLogsAndSanitizes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := testutil.OpenTestDB(t)
	svc := service.NewCategorizationRuleService(
		repository.NewCategorizationRuleRepository(g),
		repository.NewCategoryRepository(g),
	).WithBulkApply(repository.NewTransactionRepository(g), g)
	sqlDB, err := g.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	const uid int64 = 7
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), uid))
		c.Next()
	})
	handler.NewCategorizationRuleHandler(svc).Register(api)

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/apply", strings.NewReader(`{"scope":"organize"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "INTERNAL" || strings.TrimSpace(body.Error) == "" {
		t.Fatalf("body = %s, want INTERNAL with non-empty error field", w.Body.String())
	}
	for _, leak := range []string{"sql:", "SELECT", "INSERT", "UPDATE", "database is closed"} {
		if strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(leak)) {
			t.Fatalf("response leaked %q: %s", leak, w.Body.String())
		}
	}
	logText := logs.String()
	if !strings.Contains(logText, "user=7") || !strings.Contains(logText, "sql: database is closed") {
		t.Fatalf("log = %q, want user id and original error text", logText)
	}
}
