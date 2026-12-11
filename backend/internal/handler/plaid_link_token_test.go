package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

func TestCreateLinkToken_ReportsSafePlaidDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{
			name: "structured 400",
			body: `{
				"error_type":"INVALID_INPUT",
				"error_code":"INVALID_PRODUCT",
				"request_id":"HNTDNrA8F1shFEW",
				"error_message":"private-account-name",
				"display_message":"access-sandbox-fake-token",
				"documentation_url":"https://private.example/redirect",
				"suggested_action":"private-action"
			}`,
			want: "\nPlaid error: INVALID_PRODUCT\nPlaid request ID: HNTDNrA8F1shFEW",
		},
		{
			name: "unsafe code and request ID",
			body: `{
				"error_type":"INVALID_INPUT",
				"error_code":"https://private.example/redirect",
				"request_id":"access-sandbox-fake-token",
				"error_message":"private-account-name",
				"display_message":null
			}`,
			want: "\nPlaid error: INVALID_INPUT",
		},
		{
			name: "unstructured 400",
			body: `<html>private-account-name access-sandbox-fake-token</html>`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/link/token/create" {
					t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(upstream.Close)
			client, err := plaidsvc.NewSDKClient(plaidsvc.Config{
				ClientID: "fake-client", Secret: "fake-secret", Env: upstream.URL,
			})
			if err != nil {
				t.Fatal(err)
			}
			box, err := crypto.NewSecretBox(make([]byte, 32))
			if err != nil {
				t.Fatal(err)
			}
			// New Link sessions need no stored items or database reads.
			svc := plaidsvc.NewService(client, box, repository.NewPlaidItemRepository(nil), nil, nil, nil, nil, nil, nil, nil, nil)
			router := gin.New()
			handler.NewPlaidHandler(svc, "sandbox").Register(router.Group("/api/v1"))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link/token", strings.NewReader(`{"product":"transactions"}`))
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req.WithContext(auth.WithUser(req.Context(), 1)))

			var got struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			want := "Plaid couldn’t start the connection. Try again. If it still fails, share this message with your Offbook administrator." + tc.want
			if res.Code != http.StatusBadGateway || got.Code != "PLAID_UPSTREAM" || got.Error != want {
				t.Errorf("status = %d, response = %s, want 502 PLAID_UPSTREAM with %q", res.Code, res.Body, want)
			}
		})
	}
}
