package plaid_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// TestSyncTransactions_RequestsPersonalFinanceCategory asserts the wire-level
// request body sent to /transactions/sync includes
// `options.include_personal_finance_category: true`. Without this flag Plaid
// omits PFC for new items, leaving every transaction uncategorized — see #181.
func TestSyncTransactions_RequestsPersonalFinanceCategory(t *testing.T) {
	var captured map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		if err := json.Unmarshal(body, &captured); err != nil {
			t.Errorf("decode body: %v (body=%q)", err, string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"added": []any{}, "modified": []any{}, "removed": []any{},
			"next_cursor": "", "has_more": false, "request_id": "req-pfc",
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{
		ClientID: "cid",
		Secret:   "csec",
		Env:      srv.URL,
	})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if _, err := client.SyncTransactions(context.Background(), "access-sandbox-x", "", 0); err != nil {
		t.Fatalf("SyncTransactions: %v", err)
	}

	opts, ok := captured["options"].(map[string]any)
	if !ok {
		t.Fatalf("request body missing `options` block (captured=%v)", captured)
	}
	if opts["include_original_description"] != true {
		t.Error("missing original description request")
	}
	got, ok := opts["include_personal_finance_category"].(bool)
	if !ok {
		t.Fatalf("options.include_personal_finance_category missing or wrong type (options=%v)", opts)
	}
	if !got {
		t.Errorf("include_personal_finance_category = false, want true")
	}
}

func TestBankAmountPrecision(t *testing.T) {
	for _, tc := range []struct{ amount, want string }{
		{"11.250000000000000001", "11.250000000000000001"},
		{"-999999999999.999999999999999999", "-999999999999.999999999999999999"},
		{"0.0000000000000000010", "0.000000000000000001"},
		{"0", "0"}, {"0.0000000000000000001", ""}, {"1e12", ""}, {"null", ""},
	} {
		t.Run(tc.amount, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"added":[{"transaction_id":"a","account_id":"acct","date":"2026-12-02","amount":`+tc.amount+`}],"modified":[{"transaction_id":"b","account_id":"acct","date":"2026-12-02","amount":`+tc.amount+`}],"removed":[],"next_cursor":"","has_more":false,"request_id":"fixture"}`)
			}))
			defer srv.Close()
			client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "fixture", Secret: "fixture", Env: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			page, err := client.SyncTransactions(t.Context(), "fixture", "", 0)
			if err != nil || len(page.Added) != 1 || len(page.Modified) != 1 {
				t.Fatalf("sync must return both rows: %v", err)
			}
			for _, row := range []plaidsvc.PlaidTransaction{page.Added[0], page.Modified[0]} {
				mapped, err := plaidsvc.MapPlaidTransaction(row, 1, 2, 3, nil, nil)
				if tc.want == "" {
					if err == nil {
						t.Fatal("accepted missing amount or value outside ledger precision")
					}
				} else if err != nil || mapped.Amount.Neg().String() != tc.want {
					t.Fatalf("amount on %s: %v, %v", row.PlaidTransactionID, mapped.Amount, err)
				}
			}
		})
	}
}
