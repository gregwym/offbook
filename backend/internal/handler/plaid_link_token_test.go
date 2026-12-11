package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
		generic = "Plaid couldn’t start the connection. Try again. If it still fails, share this message with your Offbook administrator."
	)
	for _, tc := range []struct {
		name      string
		product   string
		mixed     bool
		responses []string
		wantError string
	}{
		{
			name:      "brokerage succeeds with Investments",
			product:   "investments",
			responses: []string{success},
		},
		{
			name:      "mixed institution requests holdings when supported",
			product:   "transactions",
			mixed:     true,
			responses: []string{success},
		},
		{
			name:      "mixed institution still rejected after dropping only Identity",
			product:   "transactions",
			mixed:     true,
			responses: []string{invalid, strings.Replace(invalid, "InitialRequest", "FinalRequest", 1)},
			wantError: "Plaid rejected the connection request even without account holder names. Share this message with your Offbook administrator.\nPlaid error: INVALID_PRODUCT\nPlaid request ID: FinalRequest",
		},
		{
			name:      "bank succeeds with Identity",
			product:   "transactions",
			responses: []string{success},
		},
		{
			name:      "bank succeeds with Transactions only",
			product:   "transactions",
			responses: []string{invalid, success},
		},
		{
			name:      "bank still rejected with Transactions only",
			product:   "transactions",
			responses: []string{invalid, strings.Replace(invalid, "InitialRequest", "FinalRequest", 1)},
			wantError: "Plaid rejected the connection request with only bank transactions. Share this message with your Offbook administrator.\nPlaid error: INVALID_PRODUCT\nPlaid request ID: FinalRequest",
		},
		{
			name:      "bank gets a different structured error",
			product:   "transactions",
			responses: []string{strings.Replace(invalid, "INVALID_PRODUCT", "INVALID_API_KEYS", 1)},
			wantError: generic + "\nPlaid error: INVALID_API_KEYS\nPlaid request ID: InitialRequest",
		},
		{
			name:      "brokerage gets INVALID_PRODUCT",
			product:   "investments",
			responses: []string{invalid},
			wantError: generic + "\nPlaid error: INVALID_PRODUCT\nPlaid request ID: InitialRequest",
		},
		{
			name:    "unsafe code and request ID",
			product: "transactions",
			responses: []string{`{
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
				if r.URL.Path == "/institutions/get_by_id" {
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if body["institution_id"] != "ins_fixture" || !reflect.DeepEqual(body["country_codes"], []any{"US"}) {
						t.Errorf("unexpected institution lookup: %#v", body)
					}
					products := []string{tc.product}
					if tc.mixed {
						products = append(products, "investments")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"institution": map[string]any{
						"institution_id": "ins_fixture", "products": products,
					}})
					return
				}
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
			req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link/token", strings.NewReader(`{"institution_id":"ins_fixture"}`))
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req.WithContext(auth.WithUser(req.Context(), 1)))
			upstream.Close()

			var got struct {
				Data struct {
					LinkToken string `json:"link_token"`
				} `json:"data"`
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if tc.wantError == "" {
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
				want := map[string]any{
					"client_name":   "Offbook",
					"language":      "en",
					"country_codes": []any{"US"},
					"user":          map[string]any{"client_user_id": "user-1"},
					"redirect_uri":  redirectURI,
					"products":      []any{tc.product},
				}
				if i == 0 && tc.product == "transactions" {
					want["optional_products"] = []any{"identity"}
				}
				if tc.product == "transactions" {
					want["transactions"] = map[string]any{"days_requested": float64(730)}
				}
				if tc.mixed {
					want["required_if_supported_products"] = []any{"investments"}
				}
				if !reflect.DeepEqual(body, want) {
					t.Errorf("attempt %d = %#v, want %#v", i+1, body, want)
				}
			}
		})
	}
}

func TestSearchInstitutions_CombinesSupportedInstitutionsByID(t *testing.T) {
	const mixed = `{"institution_id":"ins_mixed","name":"Coinbase Crypto","products":["transactions","investments","identity"]}`
	const card = `{"institution_id":"ins_card","name":"Coinbase One Card","products":["transactions"]}`
	const namesakeBank = `{"institution_id":"ins_same_bank","name":"Example","products":["transactions"]}`
	const namesakeBroker = `{"institution_id":"ins_same_broker","name":"Example","products":["investments"]}`
	calls := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string   `json:"query"`
			Products  []string `json:"products"`
			Countries []string `json:"country_codes"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/institutions/search" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.Query != "Coinbase" ||
			!reflect.DeepEqual(body.Countries, []string{"US"}) || len(body.Products) != 1 {
			t.Error("unexpected Plaid institution search")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls <- body.Products[0]
		w.Header().Set("Content-Type", "application/json")
		switch body.Products[0] {
		case "transactions":
			_, _ = io.WriteString(w, `{"institutions":[`+mixed+`,`+card+`,`+namesakeBank+`]}`)
		case "investments":
			_, _ = io.WriteString(w, `{"institutions":[`+mixed+`,`+namesakeBroker+`]}`)
		default:
			t.Errorf("unexpected search product %s", body.Products[0])
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(upstream.Close)
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "fake", Secret: "fake", Env: upstream.URL})
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := plaidsvc.NewService(client, box, repository.NewPlaidItemRepository(nil), nil, nil, nil, nil, nil, nil, nil, nil)
	api := gin.New()
	handler.NewPlaidHandler(svc, "sandbox").Register(api.Group("/api/v1"))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/institutions/search", strings.NewReader(`{"query":" Coinbase "}`))
	res := httptest.NewRecorder()
	api.ServeHTTP(res, req.WithContext(auth.WithUser(req.Context(), 1)))
	if res.Code != http.StatusOK || len(calls) != 2 {
		t.Fatalf("status=%d calls=%d body=%s", res.Code, len(calls), res.Body)
	}
	if first, second := <-calls, <-calls; first != "transactions" || second != "investments" {
		t.Fatalf("searches = %s, %s", first, second)
	}
	var got struct {
		Data []plaidsvc.Institution `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []plaidsvc.Institution{
		{ID: "ins_mixed", Name: "Coinbase Crypto", Products: []plaidsvc.LinkProduct{plaidsvc.LinkTransactions, plaidsvc.LinkInvestments}},
		{ID: "ins_card", Name: "Coinbase One Card", Products: []plaidsvc.LinkProduct{plaidsvc.LinkTransactions}},
		{ID: "ins_same_bank", Name: "Example", Products: []plaidsvc.LinkProduct{plaidsvc.LinkTransactions}},
		{ID: "ins_same_broker", Name: "Example", Products: []plaidsvc.LinkProduct{plaidsvc.LinkInvestments}},
	}
	if !reflect.DeepEqual(got.Data, want) {
		t.Fatalf("institutions = %#v, want %#v", got.Data, want)
	}
}
