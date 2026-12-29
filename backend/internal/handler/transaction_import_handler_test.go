package handler_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// These cover the handler-only branches of the AI import endpoints — the
// consent gate, the no-provider path, and job-id parsing — which short-circuit
// before any service/DB call. The extract/stage/commit logic itself is covered
// by service-layer DB tests.

// importRouter builds a router whose TransactionHandler has nil repos (the
// service is never reached on these early-return paths).
func importRouter(userID int64, reader ...*service.GlobalAISettingsService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := handler.NewTransactionHandler(service.NewTransactionService(nil, nil, nil))
	for _, settings := range reader {
		h.WithGlobalAI(settings)
	}
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), userID))
		c.Next()
	})
	h.Register(api)
	return r
}

func pdfMultipart(t *testing.T, consent bool) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, err := w.CreateFormFile("file", "stmt.pdf")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write([]byte("%PDF-1.4 fake"))
	if consent {
		_ = w.WriteField("consent", "true")
	}
	_ = w.Close()
	return &body, w.FormDataContentType()
}

func codeOf(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &env)
	return env.Code
}

func TestImportExtract_RequiresConsent(t *testing.T) {
	r := importRouter(7, service.NewGlobalAISettingsService(nil, nil))
	body, ct := pdfMultipart(t, false) // no consent
	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports?account_id=1", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if got := codeOf(t, w.Body.Bytes()); got != "IMPORT_CONSENT_REQUIRED" {
		t.Errorf("code = %q, want IMPORT_CONSENT_REQUIRED", got)
	}
}

func TestImportExtract_NoReaderIsNotImplemented(t *testing.T) {
	r := importRouter(7) // no statement reader wired
	body, ct := pdfMultipart(t, true)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports?account_id=1", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501", w.Code)
	}
	if got := codeOf(t, w.Body.Bytes()); got != "AI_IMPORT_UNAVAILABLE" {
		t.Errorf("code = %q, want AI_IMPORT_UNAVAILABLE", got)
	}
}

func TestImportCommit_InvalidJobID(t *testing.T) {
	r := importRouter(7)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports/not-a-number/commit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if got := codeOf(t, w.Body.Bytes()); got != "INVALID_REQUEST" {
		t.Errorf("code = %q, want INVALID_REQUEST", got)
	}
}

// Filters and bulk edits reject malformed input before any DB call.
func TestTransactionEndpoints_Validation(t *testing.T) {
	r := importRouter(7)
	for _, tc := range []struct {
		name, method, path, body string
	}{
		// Spending drill-down (#571): merchant only means something in the spending lens.
		{"bad spending query", http.MethodGet, "/api/v1/transactions?spending=sure", ""},
		{"merchant without spending", http.MethodGet, "/api/v1/transactions?merchant=Target", ""},
		// Bulk edit (#567): exactly one action over 1–500 ids.
		{"bulk edit without action", http.MethodPost, "/api/v1/transactions/bulk-edit", `{"ids":[1]}`},
		{"bulk edit with two actions", http.MethodPost, "/api/v1/transactions/bulk-edit", `{"ids":[1],"category_id":2,"hidden":true}`},
		{"bulk edit empty ids", http.MethodPost, "/api/v1/transactions/bulk-edit", `{"ids":[],"hidden":true}`},
		{"bulk edit malformed", http.MethodPost, "/api/v1/transactions/bulk-edit", `{"ids":"x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest || codeOf(t, w.Body.Bytes()) != "INVALID_REQUEST" {
				t.Fatalf("got %d %s", w.Code, w.Body.String())
			}
		})
	}
}
