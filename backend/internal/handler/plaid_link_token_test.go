package handler_test

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

func TestCreateLinkToken_PlaidProductFallback(t *testing.T) {
	const (
		redirectURI = "https://offbook.example/plaid/oauth-return"
		token       = "link-sandbox-test"
		success     = `{"link_token":"link-sandbox-test","expiration":"2026-12-11T20:00:00Z","request_id":"LinkRequest"}`
		invalid     = `{
			"error_type":"INVALID_INPUT",
			"error_code":"INVALID_PRODUCT",
			"request_id":"InitialRequest",
			"error_message":"private-account-name",
			"display_message":"access-sandbox-fake-token",
			"documentation_url":"https://private.example/redirect",
			"suggested_action":"private-action"
		}`
		generic  = "Plaid couldn’t start the connection. Try again. If it still fails, share this message with your Offbook administrator."
		canada   = "Canadian banks aren’t available on this Plaid account yet."
		noCredit = "This connection won’t request credit and loan details or holder names."
		noInvest = "This connection won’t request investments or holder names."
		noAddOns = "Only bank and card transactions were requested."
	)
	for _, tc := range []struct {
		name       string
		product    string
		responses  []string
		wantNotice string
		wantError  string
	}{
		{
			name:      "brokerage succeeds with Investments",
			product:   "investments",
			responses: []string{success},
		},
		// Each product step asks for US and Canada first. When that is rejected,
		// the same request for the US alone tells a Canada-only gap (the US
		// request succeeds) from a shared product gap (the next step keeps both).
		{name: "default with both consents and optional name", product: "transactions", responses: []string{success}},
		{name: "Canada rejected, US keeps both consents", product: "transactions", responses: []string{invalid, success}, wantNotice: canada},
		{name: "Canada rejected by Link customization, US keeps both consents", product: "transactions", responses: []string{strings.Replace(invalid, "INVALID_PRODUCT", "INVALID_LINK_CUSTOMIZATION", 1), success}, wantNotice: canada},
		// Missing optional holder names alone is not a warning: successful Link opens normally.
		{name: "without optional identity in both countries", product: "transactions", responses: []string{invalid, invalid, success}},
		// With optional names gone, a Canada-only gap keeps just the region notice.
		{name: "US without identity, Canada rejected", product: "transactions", responses: []string{invalid, invalid, invalid, success}, wantNotice: canada},
		{name: "without liabilities", product: "transactions", responses: []string{invalid, invalid, invalid, invalid, success}, wantNotice: noCredit},
		{name: "without investments", product: "transactions", responses: []string{invalid, invalid, invalid, invalid, invalid, invalid, success}, wantNotice: noInvest},
		{name: "transactions only", product: "transactions", responses: []string{invalid, invalid, invalid, invalid, invalid, invalid, invalid, invalid, success}, wantNotice: noAddOns},
		{
			name:      "bank still rejected with Transactions only",
			product:   "transactions",
			responses: []string{invalid, invalid, invalid, invalid, invalid, invalid, invalid, invalid, invalid, strings.Replace(invalid, "InitialRequest", "FinalRequest", 1)},
			wantError: "Plaid rejected the connection request with only bank transactions. Share this message with your Offbook administrator.\nPlaid error: INVALID_PRODUCT\nPlaid request ID: FinalRequest",
		},
		{
			name:      "bank gets a different structured error",
			product:   "transactions",
			responses: []string{invalid, strings.Replace(invalid, "INVALID_PRODUCT", "INVALID_API_KEYS", 1)},
			wantError: generic + "\nPlaid error: INVALID_API_KEYS\nPlaid request ID: InitialRequest",
		},
		{
			name:      "brokerage gets INVALID_PRODUCT",
			product:   "investments",
			responses: []string{invalid, invalid},
			wantError: generic + "\nPlaid error: INVALID_PRODUCT\nPlaid request ID: InitialRequest",
		},
		{
			name:    "unsafe code and request ID",
			product: "transactions",
			responses: []string{invalid, `{
				"error_type":"INVALID_INPUT",
				"error_code":"https://private.example/redirect",
				"request_id":"access-sandbox-fake-token",
				"error_message":"private-account-name",
				"display_message":null
			}`},
			wantError: generic + "\nPlaid error: INVALID_INPUT",
		},
		{
			name:      "unstructured 400",
			product:   "transactions",
			responses: []string{`<html>INVALID_PRODUCT private-account-name access-sandbox-fake-token</html>`},
			wantError: generic,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []map[string]any
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method != http.MethodPost || r.URL.Path != "/link/token/create" {
					t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				attempt := len(requests)
				requests = append(requests, body)
				if attempt >= len(tc.responses) {
					t.Errorf("unexpected upstream attempt %d", attempt+1)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				response := tc.responses[attempt]
				if response != success {
					w.WriteHeader(http.StatusBadRequest)
				}
				_, _ = w.Write([]byte(response))
			}))
			t.Cleanup(upstream.Close)
			client, err := plaidsvc.NewSDKClient(plaidsvc.Config{
				ClientID: "fake-client", Secret: "fake-secret", Env: upstream.URL, RedirectURI: redirectURI,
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
			req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link/token", strings.NewReader(`{"product":"`+tc.product+`"}`))
			res := httptest.NewRecorder()
			var logs bytes.Buffer
			log.SetOutput(&logs)
			router.ServeHTTP(res, req.WithContext(auth.WithUser(req.Context(), 1)))
			log.SetOutput(os.Stderr)
			upstream.Close()

			// Each rejected attempt leaves Plaid's reason in the server log.
			rejected := 0
			for _, response := range tc.responses[:len(requests)] {
				if response != success {
					rejected++
				}
			}
			if got := strings.Count(logs.String(), "plaid link token: rejected"); got != rejected {
				t.Errorf("logged %d rejected attempts, want %d:\n%s", got, rejected, logs.String())
			}
			// Plaid's free text and unchecked fields never reach the log.
			for _, private := range []string{"private-account-name", "access-sandbox-fake-token", "private.example", "private-action"} {
				if strings.Contains(logs.String(), private) {
					t.Errorf("log contains %q:\n%s", private, logs.String())
				}
			}
			if first := tc.responses[0]; strings.Contains(first, "InitialRequest") {
				var details struct {
					Code string `json:"error_code"`
				}
				_ = json.Unmarshal([]byte(first), &details)
				for _, want := range []string{"countries=[US CA]", "error_code=" + details.Code, "request_id=InitialRequest", "reason="} {
					if !strings.Contains(logs.String(), want) {
						t.Errorf("rejected attempt log lacks %q:\n%s", want, logs.String())
					}
				}
			}

			var got struct {
				Data struct {
					LinkToken string `json:"link_token"`
					Notice    string `json:"notice"`
				} `json:"data"`
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if tc.wantError == "" {
				if got.Data.Notice != tc.wantNotice {
					t.Errorf("notice = %q, want %q", got.Data.Notice, tc.wantNotice)
				}
				if res.Code != http.StatusOK || got.Data.LinkToken != token {
					t.Errorf("status = %d, response = %s, want 200 with Link token", res.Code, res.Body)
				}
			} else if res.Code != http.StatusBadGateway || got.Code != "PLAID_UPSTREAM" || got.Error != tc.wantError {
				t.Errorf("status = %d, response = %s, want 502 PLAID_UPSTREAM with %q", res.Code, res.Body, tc.wantError)
			}
			if len(requests) != len(tc.responses) {
				t.Errorf("got %d Plaid requests, want %d", len(requests), len(tc.responses))
			}
			for i, body := range requests {
				countries := []any{"US", "CA"}
				if i%2 == 1 {
					countries = []any{"US"}
				}
				step := i / 2 // product fallback step; each step tries US+CA, then US alone
				want := map[string]any{
					"client_name":   "Offbook",
					"language":      "en",
					"country_codes": countries,
					"user":          map[string]any{"client_user_id": "user-1"},
					"redirect_uri":  redirectURI,
					"products":      []any{tc.product},
				}
				if step == 0 && tc.product == "transactions" {
					want["optional_products"] = []any{"identity"}
				}
				if tc.product == "transactions" {
					want["transactions"] = map[string]any{"days_requested": float64(730)}
					switch step {
					case 0, 1:
						want["additional_consented_products"] = []any{"investments", "liabilities"}
					case 2:
						want["additional_consented_products"] = []any{"investments"}
					case 3:
						want["additional_consented_products"] = []any{"liabilities"}
					}
				}
				if !reflect.DeepEqual(body, want) {
					t.Errorf("attempt %d = %#v, want %#v", i+1, body, want)
				}
			}
		})
	}
}

func TestCreateLinkToken_RejectsUnknownOrAmbiguousRequests(t *testing.T) {
	api := gin.New()
	handler.NewPlaidHandler(nil, "sandbox").Register(api.Group("/api/v1"))
	for _, body := range []string{"{}", "{\"product\":\"statements\"}", "{\"product\":\"investments\",\"plaid_item_id\":\"old\"}"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link/token", strings.NewReader(body))
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req.WithContext(auth.WithUser(req.Context(), 1)))
		if res.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d", body, res.Code)
		}
	}
}
