package plaid_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// TestCreateLinkToken_RedirectURI asserts the wire-level /link/token/create
// body carries redirect_uri when configured (production OAuth institutions,
// #502) — for both new links and update-mode re-auth — and omits it when
// unset so sandbox doesn't need a dashboard-registered URI.
func TestCreateLinkToken_RedirectURI(t *testing.T) {
	const uri = "https://offbook.tail1234.ts.net/plaid/oauth-return"
	cases := []struct {
		name        string
		redirectURI string
		update      bool
		want        any // nil = field absent
	}{
		{"new link with redirect", uri, false, uri},
		{"update mode with redirect", uri, true, uri},
		{"new link without redirect", "", false, nil},
		{"update mode without redirect", "", true, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured map[string]any
			mux := http.NewServeMux()
			mux.HandleFunc("/link/token/create", func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
				}
				if err := json.Unmarshal(body, &captured); err != nil {
					t.Errorf("decode body: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"link_token": "link-sandbox-x", "expiration": "2026-10-20T00:00:00Z", "request_id": "req-1",
				})
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			client, err := plaidsvc.NewSDKClient(plaidsvc.Config{
				ClientID: "cid", Secret: "csec", Env: srv.URL, RedirectURI: tc.redirectURI,
			})
			if err != nil {
				t.Fatalf("client: %v", err)
			}
			if tc.update {
				_, err = client.CreateUpdateLinkToken(context.Background(), 7, "access-sandbox-x", nil)
			} else {
				_, err = client.CreateLinkToken(context.Background(), 7, plaidsvc.LinkTransactions)
			}
			if err != nil {
				t.Fatalf("create link token: %v", err)
			}
			got, present := captured["redirect_uri"]
			if tc.want == nil {
				if present {
					t.Errorf("redirect_uri = %v, want absent", got)
				}
				return
			}
			if got != tc.want {
				t.Errorf("redirect_uri = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCreateUpdateLinkToken_KeepsConsentsOnInvalidProduct(t *testing.T) {
	const accessToken = "access-sandbox-update"
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodPost || r.URL.Path != "/link/token/create" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if _, present := body["products"]; present {
			t.Error("update mode must omit products")
		}
		if _, present := body["optional_products"]; present {
			t.Error("update mode must omit optional_products")
		}
		if _, present := body["transactions"]; present {
			t.Error("update mode must omit transactions options")
		}
		if body["access_token"] != accessToken {
			t.Error("update mode must send the existing access token")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error_type":"INVALID_INPUT","error_code":"INVALID_PRODUCT","error_message":"private upstream detail","request_id":"UpdateRequest"}`))
	}))
	t.Cleanup(srv.Close)
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "test", Secret: "test", Env: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.CreateUpdateLinkToken(context.Background(), 7, accessToken, nil)
	srv.Close()
	if err == nil || !strings.HasSuffix(err.Error(), "\nPlaid error: INVALID_PRODUCT\nPlaid request ID: UpdateRequest") {
		t.Errorf("update error = %v, want safe Plaid diagnostics", err)
	}
	if requests != 2 {
		t.Errorf("got %d Plaid requests, want US+CA then US only", requests)
	}
}

// Link and institution lookups must offer Canadian institutions alongside US ones.
func TestPlaidRequests_IncludeUSAndCanada(t *testing.T) {
	countries := map[string][]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		key := r.URL.Path
		if _, update := body["access_token"]; update {
			key += " update"
		}
		countries[key], _ = body["country_codes"].([]any)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/institutions/get_by_id" {
			_, _ = w.Write([]byte(`{"institution":{"institution_id":"ins_1","name":"Bank","country_codes":["CA"],"products":[],"routing_numbers":[],"oauth":false},"request_id":"r"}`))
			return
		}
		_, _ = w.Write([]byte(`{"link_token":"link-x","expiration":"2026-10-20T00:00:00Z","request_id":"r"}`))
	}))
	t.Cleanup(srv.Close)
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "test", Secret: "test", Env: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := client.CreateLinkToken(ctx, 7, plaidsvc.LinkTransactions); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateUpdateLinkToken(ctx, 7, "access-x", nil); err != nil {
		t.Fatal(err)
	}
	if name, err := client.FetchInstitutionName(ctx, "ins_1"); err != nil || name != "Bank" {
		t.Fatalf("institution = %q, %v", name, err)
	}
	for _, key := range []string{"/link/token/create", "/link/token/create update", "/institutions/get_by_id"} {
		got := countries[key]
		if len(got) != 2 || got[0] != "US" || got[1] != "CA" {
			t.Errorf("%s country_codes = %v, want [US CA]", key, got)
		}
	}
}
